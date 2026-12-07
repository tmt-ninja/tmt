/**
 * The remote catalog's stored format: public references only (keys, pairings, credentials, drafts
 * and intents never enter it). It imports nothing, so a read-only consumer such as
 * `registered-doors` takes the format without the Remote app.
 */
export interface RemoteReference {
  readonly name: string;
  readonly kind: 'local';
  readonly url: string;
  readonly project: null;
}
export interface RemoteCatalog {
  readonly version: 1;
  readonly entries: readonly RemoteReference[];
}
export class RemoteRegistryError extends Error {
  constructor(
    readonly code:
      | 'REMOTE_SELECTOR_INVALID'
      | 'REMOTE_SELECTOR_CONFLICT'
      | 'REMOTE_SELECTOR_UNAVAILABLE',
    message: string,
  ) {
    super(message);
  }
}
export const LIMIT = 8192;
const encoder = new TextEncoder();
export function valid(
  condition: boolean,
  message = 'The remote name or link is invalid',
): asserts condition {
  if (!condition) throw new RemoteRegistryError('REMOTE_SELECTOR_INVALID', message);
}
export function fields(value: unknown, keys: readonly string[]): Record<string, unknown> {
  valid(typeof value === 'object' && value !== null && !Array.isArray(value));
  const object = value as Record<string, unknown>;
  valid(Object.keys(object).sort().join(',') === [...keys].sort().join(','));
  return object;
}
export function name(value: unknown): asserts value is string {
  valid(typeof value === 'string' && /^[a-z0-9-]{1,63}$/.test(value) && value !== 'local');
}
export function target(entry: RemoteReference): string {
  return new URL(entry.url).href;
}
export async function reference(alias: string, address: string): Promise<RemoteReference> {
  name(alias);
  valid(typeof address === 'string' && address.length <= LIMIT);
  let url: URL;
  try {
    url = new URL(address);
  } catch {
    valid(false);
  }
  valid(
    address.length <= 2048 &&
      /^https?:\/\/[A-Za-z0-9.:-]+\/[A-Za-z0-9/_-]*$/.test(address) &&
      address.endsWith('/') &&
      !url.search &&
      !url.hash &&
      !url.username &&
      !url.password,
  );
  return { name: alias, kind: 'local', url: address, project: null };
}
export async function parseCatalog(value: unknown): Promise<RemoteCatalog> {
  const row = fields(value, ['version', 'entries']);
  valid(row.version === 1 && Array.isArray(row.entries));
  valid(
    row.entries.length <= 16,
    'This browser can store at most 16 remotes. Remove one before adding another.',
  );
  const entries: RemoteReference[] = [];
  for (const raw of row.entries as unknown[]) {
    const r = fields(raw, ['name', 'kind', 'url', 'project']);
    const entry = await reference(r.name as string, r.url as string);
    valid(entry.kind === r.kind && entry.project === r.project);
    valid(!entries.some((old) => old.name === entry.name || target(old) === target(entry)));
    entries.push(Object.freeze(entry));
  }
  const catalog = { version: 1 as const, entries: Object.freeze(entries) };
  valid(
    encoder.encode(json(catalog)).length <= LIMIT,
    'The remote list is too large to store in this browser. Remove one before adding another.',
  );
  return Object.freeze(catalog);
}
export function json(catalog: RemoteCatalog): string {
  return JSON.stringify(catalog);
}
/** The catalog a stored registry value holds; `undefined` (nothing saved) is the empty catalog. */
export async function storedCatalog(raw: unknown): Promise<RemoteCatalog> {
  valid(
    raw === undefined ||
      (typeof raw === 'string' && raw.length <= LIMIT && encoder.encode(raw).length <= LIMIT),
  );
  if (raw === undefined) return { version: 1, entries: [] };
  const saved = fields(JSON.parse(raw), ['version', 'entries']);
  valid(saved.version === 1 && Array.isArray(saved.entries) && saved.entries.length <= 16);
  const entries = (saved.entries as unknown[]).filter((entry) => {
    const row = fields(entry, ['name', 'kind', 'url', 'project']);
    // Previously saved hosted references never enter a live catalog or handoff.
    return row.kind !== 'firestore';
  });
  valid(raw === JSON.stringify({ version: 1, entries: saved.entries }));
  const catalog = await parseCatalog({ version: 1, entries });
  valid(JSON.stringify({ version: 1, entries }) === json(catalog));
  return catalog;
}
