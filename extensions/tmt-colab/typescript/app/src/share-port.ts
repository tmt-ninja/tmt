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
  /** Why this page cannot be shared. */
  readonly unavailable?: 'blocks-only';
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
  keys(view, ['shared', 'workspaces'], 'goes', 'unavailable');
  requireValue(!('unavailable' in view) || view.unavailable === 'blocks-only');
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
