// The TypeScript half of the shared contract vectors (contracts/proto/vectors):
// every vector decodes through the generated descriptors, rejecting unknown
// keys, and re-encodes to the same canonical proto3 JSON, byte for byte apart
// from insignificant whitespace. go/internal/wire holds the Go half.
import { readdirSync, readFileSync } from 'node:fs';
import { fileURLToPath } from 'node:url';
import { createRegistry, fromJson, toJsonString } from '@bufbuild/protobuf';
import type { DescMethod, JsonValue } from '@bufbuild/protobuf';
import { describe, expect, it } from 'vite-plus/test';
import { file_tmt_identity_v1_identity } from '../src/gen/tmt/identity/v1/identity_pb.ts';
import { file_tmt_wire_v1_wire } from '../src/gen/tmt/wire/v1/wire_pb.ts';

const registry = createRegistry(file_tmt_identity_v1_identity, file_tmt_wire_v1_wire);
const directory = fileURLToPath(new URL('../../../../contracts/proto/vectors/', import.meta.url));
const vectors = readdirSync(directory)
  .filter((name) => name.endsWith('.json'))
  .sort()
  .map((name) => ({ name, raw: readFileSync(directory + name, 'utf8') }));

// The vector's bytes without insignificant whitespace: field order, spelling
// and any duplicate key survive, unlike a parse and re-stringify.
function compact(raw: string): string {
  let out = '';
  let inString = false;
  for (let i = 0; i < raw.length; i++) {
    const c = raw[i];
    if (inString) {
      out += c;
      if (c === '\\') out += raw[++i];
      else if (c === '"') inString = false;
    } else if (c === '"') {
      inString = true;
      out += c;
    } else if (!' \t\n\r'.includes(c)) out += c;
  }
  return out;
}

// What the generated codec writes for the vector's request and response.
function reencoded(vector: Record<string, JsonValue>): string {
  const descriptor = method(vector.method as string);
  const request = toJsonString(descriptor.input, fromJson(descriptor.input, vector.request));
  const response = toJsonString(descriptor.output, fromJson(descriptor.output, vector.response));
  return `{"method":${JSON.stringify(vector.method)},"request":${request},"response":${response}}`;
}

function method(name: string): DescMethod {
  const [service, rpc] = name.split('/');
  const found = registry.getService(service)?.methods.find((m) => m.name === rpc);
  if (!found) throw new Error(`No generated method ${name}.`);
  return found;
}

describe('contract vectors', () => {
  it('cover every generated method', () => {
    expect(vectors.length).toBeGreaterThan(0);
    const named = new Set(vectors.map(({ raw }) => (JSON.parse(raw) as { method: string }).method));
    const generated = [file_tmt_identity_v1_identity, file_tmt_wire_v1_wire].flatMap((file) =>
      file.services.flatMap((service) =>
        service.methods.map((m) => `${service.typeName}/${m.name}`),
      ),
    );
    expect(generated.filter((name) => !named.has(name))).toEqual([]);
  });

  it.each(vectors)('$name round-trips through the generated messages', ({ raw }) => {
    const vector = JSON.parse(raw) as Record<string, JsonValue>;
    expect(Object.keys(vector)).toEqual(['method', 'request', 'response']);
    expect(compact(raw)).toBe(reencoded(vector));
  });

  it('refuses a vector whose bytes the codec would not write (negative control)', () => {
    // A duplicate key and an exponent spelling both parse to the canonical
    // value, so only a comparison of the original bytes catches them.
    for (const raw of [
      '{"method":"tmt.wire.v1.WireService/Info","request":{},"response":{"wire":9,"wire":1,"minPeer":1}}',
      '{"method":"tmt.wire.v1.WireService/Info","request":{},"response":{"wire":1e0,"minPeer":1}}',
    ]) {
      expect(compact(raw)).not.toBe(reencoded(JSON.parse(raw) as Record<string, JsonValue>));
    }
  });
});
