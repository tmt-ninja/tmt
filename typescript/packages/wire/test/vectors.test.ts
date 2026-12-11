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
    expect(Object.keys(vector).sort()).toEqual(['method', 'request', 'response']);
    const descriptor = method(vector.method as string);
    for (const [side, schema] of [
      ['request', descriptor.input],
      ['response', descriptor.output],
    ] as const) {
      const message = fromJson(schema, vector[side]);
      expect(toJsonString(schema, message), side).toBe(JSON.stringify(vector[side]));
    }
  });
});
