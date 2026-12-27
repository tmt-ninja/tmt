/** Code of the app did not come: Colab stopped, or an upgrade took the file away. */
export class CodeUnavailableError extends Error {
  constructor(
    cause: unknown,
    /** Which code. */
    readonly part: string,
  ) {
    super('Page code unavailable', { cause });
  }
}

const RELOADED = 'colab-code-reload';
const reloads = () => {
  try {
    return globalThis.sessionStorage;
  } catch {
    return undefined;
  }
};
/** Whether a reload was tried already and this code still did not come: the next one is the person's.
 * Each part has its own mark, as the blocks can come where another part does not. */
export const codeReloaded = ({ part }: CodeUnavailableError) =>
  reloads()?.getItem(`${RELOADED}:${part}`) !== null;
/** Chromium keeps a failed import until the page reloads, and an upgrade gives the file a new name. */
export function reloadForCode({ part }: CodeUnavailableError): void {
  reloads()?.setItem(`${RELOADED}:${part}`, 'tried');
  location.reload();
}
/** Code that a route needs. When it does not come, the route's failure card waits until Colab answers;
 * the router's own lazy components reload the tab at once, also while nothing answers. */
export const lateCode = <T>(part: string, code: Promise<T>): Promise<T> =>
  code.then(
    (value) => {
      reloads()?.removeItem(`${RELOADED}:${part}`);
      return value;
    },
    (error: unknown) => {
      throw new CodeUnavailableError(error, part);
    },
  );
