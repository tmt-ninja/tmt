/** Test-only Yjs encoders; production foreign decoding remains in Worker. */
import * as Y from 'yjs';
/** Make a source update against the exact fixture structs. An offset inserts instead of replacing. */
export function pageUpdate(source: string, base?: Uint8Array, offset?: number): Uint8Array {
  const doc = new Y.Doc();
  try {
    if (base) Y.applyUpdate(doc, base);
    const seen = Y.encodeStateVector(doc);
    const html = doc.getText('html');
    if (offset === undefined && html.length) html.delete(0, html.length);
    html.insert(offset ?? 0, source);
    return Y.encodeStateAsUpdate(doc, seen);
  } finally {
    doc.destroy();
  }
}

export function invalidUpdates(): Uint8Array[] {
  const unknown = new Y.Doc();
  unknown.getText('permission').insert(0, 'editor');
  const rich = new Y.Doc();
  rich.getText('html').insert(0, 'formatted', { bold: true });
  const nested = new Y.Doc();
  nested.getMap('meta').set('title', new Y.Map());
  const mixed = new Y.Doc();
  mixed.getMap('html').set('not-text', 'value');
  return [unknown, rich, nested, mixed].map((doc) => {
    const bytes = Y.encodeStateAsUpdate(doc);
    doc.destroy();
    return bytes;
  });
}

/** A plain metadata seed for real Worker preservation/refusal scenarios. */
export function metadataUpdate(metadata: Record<string, unknown>): Uint8Array {
  const doc = new Y.Doc();
  try {
    doc.getText('html').insert(0, '<p>Registered page</p>');
    const meta = doc.getMap('meta');
    meta.set('title', 'Registered page');
    for (const [key, value] of Object.entries(metadata)) meta.set(key, value);
    return Y.encodeStateAsUpdate(doc);
  } finally {
    doc.destroy();
  }
}
