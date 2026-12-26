import { CodeUnavailableError } from './code-unavailable.js';

/** The blocks' parts and editor, which load only for a page that has blocks (#6005). */
type BlocksCode = typeof import('./structured-page-live.js');

let loading: Promise<BlocksCode> | undefined;

export function loadBlocks(): Promise<BlocksCode> {
  return (loading ??= import('./structured-page-live.js').then(
    (code) => {
      reloads()?.removeItem(RELOADED);
      return code;
    },
    (error: unknown) => {
      loading = undefined;
      throw new CodeUnavailableError(error);
    },
  ));
}

const RELOADED = 'colab-code-reload';
const reloads = () => {
  try {
    return globalThis.sessionStorage;
  } catch {
    return undefined;
  }
};
/** Whether a reload was tried already and the code still did not come: the next one is the person's. */
export const codeReloaded = () => (reloads() ? reloads()!.getItem(RELOADED) !== null : true);
/** Chromium keeps a failed import until the page reloads, and an upgrade gives the file a new name. */
export function reloadForCode(): void {
  reloads()?.setItem(RELOADED, 'tried');
  location.reload();
}
