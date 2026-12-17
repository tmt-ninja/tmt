import ReactDefault, * as React from 'react';
import ReactDOM, * as ReactDOMExports from 'react-dom';
import * as jsxRuntime from 'react/jsx-runtime';
import { createRoot } from 'react-dom/client';
import htm from 'htm';
import { icons } from '../icons.js';
import { installScopePortals } from '../ds-scope.js';
import { libraries, sharedParts, ui } from '../entry.js';
import { sha256Hex } from '../../sha256.js';

type WorkPage = {
  title: string;
  href: string;
  summary?: string;
  projects?: readonly string[];
  stage?: string;
  owner?: string;
  needsYou?: boolean;
  updated?: string;
};
const workPages = new Map<string, WorkPage | null>();
const workListeners = new Set<() => void>();
const subscribeWork = (listener: () => void) => {
  workListeners.add(listener);
  return () => {
    workListeners.delete(listener);
  };
};
function useWorkPage(page: string): WorkPage | null | undefined {
  return React.useSyncExternalStore(
    subscribeWork,
    () => (registerBlockData ? workPages.get(page) : null),
    () => null,
  );
}
type BlockData = { type: 'work-bundle'; page: string; data: WorkPage | null };
const registerBlockData = (
  window as Window & { __colabBlockData?: (sink: (value: BlockData) => void) => void }
).__colabBlockData;
registerBlockData?.((value) => {
  if (
    value.type === 'work-bundle' &&
    typeof value.page === 'string' &&
    value.page.length <= 128 &&
    (value.data === null ||
      (value.data && typeof value.data.title === 'string' && typeof value.data.href === 'string'))
  ) {
    workPages.set(value.page, value.data);
    workListeners.forEach((listener) => listener());
  }
});
const modules = Object.freeze({
  react: Object.freeze({ ...React, default: ReactDefault }),
  'react-dom': Object.freeze({ ...ReactDOMExports, default: ReactDOM }),
  'react/jsx-runtime': Object.freeze({ ...jsxRuntime, default: jsxRuntime }),
});

/** The peer modules a library may be given (#8033): installed libraries, one instance each. */
const PEERS = new Set(['@emotion/react', '@emotion/styled']);

/** The actual opaque frame or standalone verifies the stored bytes before adding a classic script.
 * `peers` are the frame's installed peer libraries by package, added to React's modules. */
function loadLibrary(
  script: string,
  digest: string,
  peers: Readonly<Record<string, object>> = {},
): object | undefined {
  if (sha256Hex(new TextEncoder().encode(script)) !== digest) return;
  if (Object.keys(peers).some((name) => !PEERS.has(name))) return;
  const element = document.createElement('script') as HTMLScriptElement & {
    tmtModules?: Readonly<Record<string, object>>;
    tmtLibrary?: unknown;
  };
  element.tmtModules = Object.keys(peers).length
    ? Object.freeze({ ...modules, ...peers })
    : modules;
  element.textContent =
    'try{document.currentScript.tmtLibrary=' +
    script +
    '(document.currentScript.tmtModules);}catch{}';
  document.head.append(element);
  element.remove();
  const library = element.tmtLibrary;
  if (library && typeof library === 'object') return Object.freeze(library);
}

/**
 * The `react` page-runtime chunk (#1693, #6077): what a page that asks for React, or one whose
 * design-system components run on it, finds on `window.tmt`, with no network and no build step.
 * `html` is htm bound to React, so a page writes components as tagged templates instead of JSX.
 * `ui` and `sharedParts` are the base's registry, which the later chunks fill before the seal.
 */
const runtime = Object.freeze({
  React,
  createRoot,
  html: htm.bind(React.createElement),
  icons,
  libraries,
  loadLibrary,
  sharedParts,
  sharedData: Object.freeze({ page: useWorkPage }),
  ui,
});
Object.defineProperty(window, 'tmt', { value: runtime, enumerable: true });

// Component scopes can be present in the initial page or inserted by the page later.
if (typeof document !== 'undefined') installScopePortals(document);
