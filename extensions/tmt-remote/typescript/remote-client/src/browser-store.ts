/** Private origin-local opener. Public registry APIs never expose the device record. */
export function request<T>(open: () => IDBRequest<T>): Promise<T> {
  return new Promise((resolve, reject) => {
    const pending = open();
    pending.onsuccess = () => resolve(pending.result);
    pending.onerror = () => reject(pending.error ?? new Error('Device storage failed.'));
  });
}
async function openDevice(): Promise<IDBDatabase> {
  const opening = indexedDB.open('tmt-remote', 1);
  opening.onupgradeneeded = () => opening.result.createObjectStore('device');
  return request(() => opening);
}
export async function deviceObjects(mode: IDBTransactionMode): Promise<IDBObjectStore> {
  return (await openDevice()).transaction('device', mode).objectStore('device');
}
/** One device-store transaction; the connection is closed when it ends, on success or failure. */
async function withDevice<T>(
  mode: IDBTransactionMode,
  use: (objects: IDBObjectStore) => Promise<T>,
): Promise<T> {
  const database = await openDevice();
  try {
    return await use(database.transaction('device', mode).objectStore('device'));
  } finally {
    database.close();
  }
}
export function readDevice(key: string): Promise<unknown> {
  return withDevice('readonly', (objects) => request(() => objects.get(key)));
}
/** Resolves once the transaction commits, so a reported save is durable. */
export function writeDevice(key: string, value: unknown): Promise<void> {
  return withDevice(
    'readwrite',
    (objects) =>
      new Promise<void>((resolve, reject) => {
        const transaction = objects.transaction;
        transaction.oncomplete = () => resolve();
        transaction.onabort = transaction.onerror = () =>
          reject(transaction.error ?? new Error('Device storage failed.'));
        objects.put(value, key);
      }),
  );
}
const REGISTRY = 'remotes-v1';
/**
 * Read the registry without ever creating or changing this browser's store (#7354): open with no
 * version, so an existing store never upgrades, and abort the upgrade a missing store would run, so
 * none is left behind. One readonly get; `undefined` when nothing is saved.
 */
export function peekRegistry(): Promise<unknown> {
  return new Promise((resolve, reject) => {
    const opening = indexedDB.open('tmt-remote');
    opening.onupgradeneeded = () => opening.transaction!.abort();
    opening.onblocked = () => reject(new Error('Device storage is blocked.'));
    opening.onerror = () => reject(opening.error ?? new Error('Device storage failed.'));
    opening.onsuccess = () => {
      const database = opening.result;
      try {
        if (!database.objectStoreNames.contains('device')) return resolve(undefined);
        const reading = database.transaction('device', 'readonly').objectStore('device');
        request(() => reading.get(REGISTRY)).then(resolve, reject);
      } catch (error) {
        reject(error);
      } finally {
        database.close();
      }
    };
  });
}
export async function readRegistry(): Promise<unknown> {
  const objects = await deviceObjects('readonly');
  try {
    return await request(() => objects.get(REGISTRY));
  } finally {
    objects.transaction.db.close();
  }
}
/** Compare and replace one public key atomically; no retry, clear or device access. */
export async function writeRegistry(expected: unknown, text: string): Promise<void> {
  const objects = await deviceObjects('readwrite');
  const transaction = objects.transaction;
  await new Promise<void>((resolve, reject) => {
    let conflict = false;
    transaction.oncomplete = () => resolve();
    transaction.onabort = transaction.onerror = () =>
      reject(new Error(conflict ? 'Registry changed' : 'Registry unavailable'));
    const read = objects.get(REGISTRY);
    read.onsuccess = () => {
      if (read.result !== expected) {
        conflict = true;
        transaction.abort();
      } else objects.put(text, REGISTRY);
    };
  }).finally(() => transaction.db.close());
}
