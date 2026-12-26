import { exactKeys, generatedId, requireValue } from '@tmt/colab-client';

/** One way into a shared page. The serve keeps its secret: this names it only. */
export interface ShareAddress {
  readonly id: string;
  readonly right: 'edit' | 'view';
  readonly client: 'browser' | 'mcp';
  /** The name on the comments of an MCP client. */
  readonly name?: string;
}
export interface ShareWorkspace {
  readonly name: string;
  readonly address: string;
  readonly default: boolean;
}
export interface ShareView {
  readonly shared: {
    readonly workspace: string;
    /** Whether the workspace answered just now. Without it nothing can be changed. */
    readonly reachable: boolean;
    /** None are left after a stop that could not finish: the page is still there, closed. */
    readonly addresses: readonly ShareAddress[];
  } | null;
  readonly workspaces: readonly ShareWorkspace[];
  /** What sharing would copy, beside the page's text. */
  readonly goes?: {
    readonly pictures: number;
    readonly files: number;
    readonly bytes: number;
    /** The names of files that a block shows and that are not here. */
    readonly missing: readonly string[];
  };
  /** What goes on with this page now, begun by an earlier request. */
  readonly working?: 'start' | 'stop';
  /** Why this page cannot be shared. */
  readonly unavailable?: 'blocks-only' | 'board';
}
/** Each change answers the state after it (#8980). */
export interface SharePort {
  read(page: string, signal?: AbortSignal): Promise<ShareView>;
  start(page: string, workspace: string): Promise<ShareView>;
  add(page: string, address: Omit<ShareAddress, 'id'>): Promise<ShareView>;
  /** The whole address, with its secret, for the person who asked for it. */
  copy(page: string, address: string): Promise<string>;
  end(page: string, address: string): Promise<ShareView>;
  stop(page: string): Promise<{ view: ShareView } & ShareHome>;
}
/** Where a shared page came home to, if not into its own page alone: IDs of new pages. */
export interface ShareHome {
  /** The text, if it could not go back into its page. */
  readonly saved?: string;
  /** The comments, if they did not fit beside the text. */
  readonly comments?: readonly string[];
  /** An earlier share of the page, left by the owner, did not end: its service does not answer. */
  readonly unconfirmed?: boolean;
}
/** The serve refused, so nothing changed. Any other failure leaves the result open. */
export class ShareRefused extends Error {
  constructor(readonly code = '') {
    super(code);
  }
}

const keys = (value: Record<string, unknown>, required: string[], ...optional: string[]) =>
  exactKeys(value, [...required, ...optional.filter((key) => key in value)]);

export function shareView(value: unknown): ShareView {
  requireValue(value !== null && typeof value === 'object');
  const view = value as Record<string, any>;
  keys(view, ['shared', 'workspaces'], 'goes', 'unavailable', 'working');
  requireValue(!('working' in view) || ['start', 'stop'].includes(view.working));
  requireValue(!('unavailable' in view) || ['blocks-only', 'board'].includes(view.unavailable));
  if ('goes' in view) {
    exactKeys(view.goes, ['pictures', 'files', 'bytes', 'missing']);
    const { pictures, files, bytes, missing } = view.goes;
    requireValue(
      [pictures, files, bytes].every(
        (count) => Number.isSafeInteger(count) && Number(count) >= 0,
      ) &&
        Array.isArray(missing) &&
        missing.every((name) => typeof name === 'string'),
    );
  }
  requireValue(Array.isArray(view.workspaces));
  for (const workspace of view.workspaces) {
    exactKeys(workspace, ['name', 'address', 'default']);
    requireValue(
      typeof workspace.name === 'string' &&
        typeof workspace.address === 'string' &&
        typeof workspace.default === 'boolean',
    );
  }
  if (view.shared !== null) {
    exactKeys(view.shared, ['workspace', 'reachable', 'addresses']);
    const { workspace, reachable, addresses } = view.shared;
    requireValue(
      typeof workspace === 'string' && typeof reachable === 'boolean' && Array.isArray(addresses),
    );
    for (const address of addresses) {
      keys(address, ['id', 'right', 'client'], 'name');
      generatedId(address.id);
      requireValue(
        ['edit', 'view'].includes(address.right) &&
          ['browser', 'mcp'].includes(address.client) &&
          (!('name' in address) || typeof address.name === 'string'),
      );
    }
  }
  return view as ShareView;
}

export type ShareOperation = `share.${'read' | 'start' | 'address' | 'copy' | 'end' | 'stop'}`;

/** What the serve does for sharing a page by address (#8980), each a signed request. */
export function shareClient(
  signed: (
    page: string,
    operation: ShareOperation,
    payload: object,
  ) => Promise<Record<string, any>>,
): SharePort {
  /** The serve answers with the page's sharing as it is after the request. */
  async function ask(
    page: string,
    operation: ShareOperation,
    payload: object,
    keys: string[] = ['share'],
  ): Promise<Record<string, any>> {
    try {
      const answer = await signed(page, operation, payload);
      exactKeys(answer, [
        'operationId',
        ...keys,
        ...['saved', 'comments', 'address', 'earlier', 'unconfirmed'].filter(
          (key) => key in answer,
        ),
      ]);
      return answer;
    } catch (error) {
      // A `ManagementError`.
      const { code } = error as { code?: unknown };
      if (
        typeof code === 'string' &&
        !['UNKNOWN', 'UNAVAILABLE', 'COLAB_SHARE_UNREACHABLE'].includes(code)
      )
        throw new ShareRefused(code);
      throw error;
    }
  }
  return {
    read: async (page) => shareView((await ask(page, 'share.read', {})).share),
    start: async (page, workspace) =>
      shareView((await ask(page, 'share.start', { workspace })).share),
    add: async (page, address) => shareView((await ask(page, 'share.address', address)).share),
    copy: async (page, address) => {
      const { url } = await ask(page, 'share.copy', { address }, ['url']);
      requireValue(typeof url === 'string' && /^http:\/\/(127\.0\.0\.1|localhost):/.test(url));
      return url;
    },
    end: async (page, address) => shareView((await ask(page, 'share.end', { address })).share),
    stop: async (page) => {
      const { share, saved, comments, unconfirmed } = await ask(page, 'share.stop', {});
      if (saved !== undefined) generatedId(saved);
      if (comments !== undefined) {
        requireValue(Array.isArray(comments) && comments.length > 0);
        comments.forEach((id: string) => generatedId(id));
      }
      return { view: shareView(share), saved, comments, unconfirmed };
    },
  };
}
