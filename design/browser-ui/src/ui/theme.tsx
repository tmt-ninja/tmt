import { useContext, useLayoutEffect, useState, type ReactNode } from 'react';
import {
  PortalContainer,
  Scope,
  findDomScope,
  scopePortal,
  useDsScope,
  type ScopeValue,
} from './scope.js';
export { DsScope, useDsScope } from './scope.js';

export type UiThemeMode = 'light' | 'dark' | 'system';

/** The document's one host for layers outside a design stage: the body's last child, after the
 * product's chrome. A layer drawn inside the content it came from paints under chrome that shares
 * its z-index and comes later in the document, such as a side panel (#7193). */
function layerHost(document: Document): HTMLElement {
  const found = document.body.querySelector<HTMLElement>(':scope > [data-tmt-ui-layers]');
  if (found) return found;
  const host = document.createElement('div');
  host.setAttribute('data-tmt-ui-layers', '');
  document.body.append(host);
  return host;
}

/** Where an island outside a design stage draws its layers. Inside a native dialog or popover, which
 * the browser puts in its top layer and which makes the rest of the page inert, the island keeps them
 * in its own wrapper, in that top layer; elsewhere they go to the document's layer host. */
function layerPlace(node: HTMLElement): HTMLElement | 'island' {
  return node.closest('dialog, [popover]') ? 'island' : layerHost(node.ownerDocument);
}

/** A local variable/utility namespace. Never sets document or body theme. Without `theme` it
 * follows the host's own tokens (`--tmt-ui-*`), so a block on a page a person set dark is dark
 * whatever the system's setting (#6749); with no host tokens that is the system's theme. Its
 * layers draw in the design stage's portal inside a stage, in the island inside a native dialog or
 * popover, else in the document's layer host, where they take the document's host tokens. */
export function UiTheme({ theme, children }: { theme?: UiThemeMode; children: ReactNode }) {
  const [container, setContainer] = useState<HTMLDivElement | null>(null);
  const [node, setNode] = useState<HTMLDivElement | null>(null);
  const [domScope, setDomScope] = useState<ScopeValue>();
  const [place, setPlace] = useState<HTMLElement | 'island' | null>(null);
  const inherited = useDsScope();
  useLayoutEffect(() => {
    if (!node || inherited) return;
    const found = findDomScope(node);
    setDomScope(found);
    if (!found) setPlace(layerPlace(node));
    // A dynamically inserted page scope may not have its runtime-owned portal yet.
    if (!found?.root || found.portal) return;
    const observer = new MutationObserver(() => {
      const current = findDomScope(node);
      if (current?.portal) {
        setDomScope(current);
        observer.disconnect();
      }
    });
    observer.observe(found.root, { childList: true });
    return () => observer.disconnect();
  }, [node, inherited]);
  const scope = inherited ?? domScope;
  const portal =
    scope && (!scope.portal || !container || !scope.portal.contains(container)) ? null : container;
  return (
    <div data-tmt-ui="" data-tmt-theme={theme} ref={setNode}>
      <Scope.Provider value={scope}>
        <PortalContainer.Provider value={portal}>
          {children}
          {scope ? (
            scope.portal &&
            scopePortal(
              <div
                data-tmt-ui=""
                data-tmt-theme={theme}
                data-tmt-ds-theme-portal=""
                ref={setContainer}
              />,
              scope.portal,
            )
          ) : place === 'island' ? (
            <div data-tmt-ui-portal="" ref={setContainer} />
          ) : (
            place &&
            scopePortal(
              <div
                data-tmt-ui=""
                data-tmt-theme={theme}
                data-tmt-ui-portal=""
                ref={setContainer}
              />,
              place,
            )
          )}
        </PortalContainer.Provider>
      </Scope.Provider>
    </div>
  );
}

/** Pass this to Radix Portal.container; wait for non-null, never fall back to body. */
export function useUiPortalContainer(): HTMLElement | null {
  const container = useContext(PortalContainer);
  if (container === undefined) throw new Error('UI portals require an originating UiTheme');
  return container;
}
