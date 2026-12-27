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
  /** Runs outside this computer, with limits of its own. */
  readonly hosted?: true;
}
/** What a person gives to others: a hosted service takes an agent's secret in a header, not in the address. */
export interface ShareCopy {
  readonly url: string;
  readonly bearer?: string;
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
    /** The page as a hosted workspace counts it, and the most it takes. With such a workspace only. */
    readonly text?: number;
    readonly hostedText?: number;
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
  /** The whole address, with its secret, for the person who asked for it. It is on this computer, or at
   * `hosted`, the address of the page's workspace. */
  copy(page: string, address: string, hosted?: string): Promise<ShareCopy>;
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
  /** All is home, and the service still has a copy that nobody can open. */
  readonly undeleted?: boolean;
}
/** The serve refused, so nothing changed. Any other failure leaves the result open. */
export class ShareRefused extends Error {
  constructor(readonly code = '') {
    super(code);
  }
}

const keys = (value: Record<string, unknown>, required: string[], ...optional: string[]) =>
  exactKeys(value, [...required, ...optional.filter((key) => key in value)]);

/** Where a shared page is, if its workspace runs outside this computer. */
export const hostedAt = ({ shared, workspaces }: ShareView) =>
  workspaces.find((one) => one.hosted && one.name === shared?.workspace)?.address;

export function shareView(value: unknown): ShareView {
  requireValue(value !== null && typeof value === 'object');
  const view = value as Record<string, any>;
  keys(view, ['shared', 'workspaces'], 'goes', 'unavailable', 'working');
  requireValue(!('working' in view) || ['start', 'stop'].includes(view.working));
  requireValue(!('unavailable' in view) || ['blocks-only', 'board'].includes(view.unavailable));
  if ('goes' in view) {
    keys(view.goes, ['pictures', 'files', 'bytes', 'missing'], 'text', 'hostedText');
    const { pictures, files, bytes, missing, text = 0, hostedText = 0 } = view.goes;
    requireValue(
      'text' in view.goes === 'hostedText' in view.goes &&
        [pictures, files, bytes, text, hostedText].every(
          (count) => Number.isSafeInteger(count) && Number(count) >= 0,
        ) &&
        Array.isArray(missing) &&
        missing.every((name) => typeof name === 'string'),
    );
  }
  requireValue(Array.isArray(view.workspaces));
  for (const workspace of view.workspaces) {
    keys(workspace, ['name', 'address', 'default'], 'hosted');
    requireValue(
      typeof workspace.name === 'string' &&
        typeof workspace.address === 'string' &&
        typeof workspace.default === 'boolean' &&
        (!('hosted' in workspace) || workspace.hosted === true),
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
        ...['saved', 'comments', 'address', 'earlier', 'unconfirmed', 'undeleted', 'bearer'].filter(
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
    copy: async (page, address, hosted) => {
      const { url, bearer } = await ask(page, 'share.copy', { address }, ['url']);
      requireValue(
        typeof url === 'string' &&
          (hosted
            ? url.startsWith('https://') && new URL(url).origin === hosted
            : /^http:\/\/(127\.0\.0\.1|localhost):/.test(url)),
      );
      requireValue(bearer === undefined || (!!hosted && /^[\w-]{43}$/.test(bearer)));
      return { url, bearer };
    },
    end: async (page, address) => shareView((await ask(page, 'share.end', { address })).share),
    stop: async (page) => {
      const { share, saved, comments, unconfirmed, undeleted } = await ask(page, 'share.stop', {});
      if (saved !== undefined) generatedId(saved);
      if (comments !== undefined) {
        requireValue(Array.isArray(comments) && comments.length > 0);
        comments.forEach((id: string) => generatedId(id));
      }
      return { view: shareView(share), saved, comments, unconfirmed, undeleted };
    },
  };
}
