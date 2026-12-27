/** The waits before a stylesheet that failed is asked for again. The first is none: Safari that was
 * closed and opened again answers the first request with a refusal from before the page's session. */
export const SHEET_RETRY_MS = [0, 1_000, 3_000, 8_000];

export type ModuleSheet = {
  /** The link in the document now; a retry puts a new one in its place. */
  readonly link: HTMLLinkElement;
  /** Settles once the sheet applies, or rejects when the last retry failed too. */
  readonly ready: Promise<void>;
  remove(): void;
};

/**
 * Link one stylesheet and keep asking for it. The browser reports a sheet that did not arrive only
 * to the link itself, so without this a page is drawn bare and stays so (#8762). `loaded` runs on
 * each load, before `ready` settles.
 */
export function linkSheet(href: string, loaded: () => void): ModuleSheet {
  let removed = false;
  let timer: ReturnType<typeof setTimeout> | undefined;
  let link: HTMLLinkElement;
  let settle!: { resolve(): void; reject(error: Error): void };
  const ready = new Promise<void>((resolve, reject) => (settle = { resolve, reject }));
  // A user that only needs the styles sooner or later (the search) does not wait for them.
  ready.catch(() => {});
  const place = (attempt: number) => {
    const next = document.createElement('link');
    next.rel = 'stylesheet';
    next.href = href;
    next.onload = () => {
      loaded();
      settle.resolve();
    };
    next.onerror = () => {
      if (removed) return;
      const wait = SHEET_RETRY_MS[attempt];
      if (wait === undefined) return settle.reject(new Error('Page styles unavailable'));
      timer = setTimeout(() => place(attempt + 1), wait);
    };
    if (attempt) link.replaceWith(next);
    else document.head.append(next);
    link = next;
  };
  place(0);
  return {
    get link() {
      return link;
    },
    ready,
    remove() {
      removed = true;
      clearTimeout(timer);
      link.remove();
      // Nobody is left to wait for it.
      settle.resolve();
    },
  };
}
