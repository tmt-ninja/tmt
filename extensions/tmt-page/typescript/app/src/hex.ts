import { digest } from '@tmt/colab-client';

export function hex(bytes: Uint8Array): string {
  return [...bytes].map((byte) => byte.toString(16).padStart(2, '0')).join('');
}

/** The `sha256` that names a file's bytes, in an export's manifest and in what a visitor sends. */
export async function attachmentDigest(bytes: Uint8Array): Promise<string> {
  return hex(await digest(bytes));
}
