#!/bin/sh
# Regenerate the pinned web renderer from the workspace's Rust toolchain and bindgen.
set -eu

# Capture the original wire bytes for the TypeScript renderer. Use a checkout
# with the Rust vector and released web asset, even after the crate is retired.
if [ "${1:-}" = --record-fixture ]; then
  [ "$#" -eq 3 ] || { echo 'usage: --record-fixture <rust-checkout> <output.json>' >&2; exit 2; }
  node --input-type=module - "$2" "$3" <<'NODE'
// Record only from the frozen Rust web build, never from the implementation under test.
import assert from 'node:assert/strict';
import { createHash } from 'node:crypto';
import { readFileSync, writeFileSync } from 'node:fs';
import { resolve } from 'node:path';
import { pathToFileURL } from 'node:url';
const [checkout, output] = process.argv.slice(2);
const dir = resolve(checkout, 'extensions/tmt-colab/typescript/app/terminal-frame-assets');
const vector = JSON.parse(
  readFileSync(resolve(checkout, 'rust/crates/tmt-tui-wasm/tests/vectors/v1.json'), 'utf8'),
);
const wasm = readFileSync(resolve(dir, 'tmt_tui_wasm_bg.wasm'));
const hash = (b) => createHash('sha256').update(b).digest('hex');
const sha = hash(wasm);
assert.equal(sha, 'a6c09de9acd9bdddcffd67fa677339d0189bf4b901dcd7028983b7123c7cc353');
const api = await import(pathToFileURL(resolve(dir, 'tmt_tui_wasm.js')));
api.initSync({ module: wasm });
const registry = api.registry();
assert.deepEqual(JSON.parse(registry), vector.registry);
const cases = [];
const raw = [];
function record(name, input) {
  let value,
    error = false;
  try {
    value = api.render(input.component, input.props_json, input.width, input.height);
  } catch (e) {
    value = String(e);
    error = true;
  }
  raw.push({ name, input, error, output: value });
  if (error) {
    cases.push({ name, input, error: value });
    return;
  }
  const { cells, ...grid } = JSON.parse(value);
  const cells_rle = [];
  for (const cell of cells) {
    const prev = cells_rle.at(-1);
    if (prev && JSON.stringify(prev[1]) === JSON.stringify(cell)) prev[0]++;
    else cells_rle.push([1, cell]);
  }
  cases.push({ name, input, ok: { ...grid, cells_rle } });
}
for (const c of vector.cases) record(c.name, c.input);
for (const component of vector.registry.components) {
  const input = vector.cases.find((c) => c.input.component === component && c.expected.ok).input;
  record(component + '-tiny', { ...input, width: 3, height: 1 });
  record(component + '-roomy', { ...input, width: 80, height: 4 });
}
const rawSha256 = hash(JSON.stringify({ registry, cases: raw }) + '\n');
assert.equal(rawSha256, '482f5e47f0801e0e4444298a4fdf3194ec4afebf725f94cfc1df91e28b8b27fc');
const provenance = {
  source: 'rust/crates/tmt-tui-wasm',
  checkout: 'f742757235b4c461417477e249a9ce7fb7769338',
  rendererCommit: '4684497adf79a524c2429cc7be2611e8738230b9',
  wasmSha256: sha,
  rawSha256,
  command:
    'sh extensions/tmt-colab/scripts/terminal-frame-regen.sh --record-fixture <f742757235-checkout> <output.json>',
};
writeFileSync(output, JSON.stringify({ provenance, registry, cases }, null, 2) + '\n');
NODE
  exit 0
fi

root=$(CDPATH= cd -- "$(dirname "$0")/../../.." && pwd -P)
out=${1:-"$root/extensions/tmt-colab/typescript/app/terminal-frame-assets"}
mkdir -p "$out"
out=$(CDPATH= cd -- "$out" && pwd -P)
tmp=$(mktemp -d "${TMPDIR:-/tmp}/colab-terminal-regen.XXXXXX")
trap 'rm -rf "$tmp"' EXIT HUP INT TERM
test "$(wasm-bindgen --version)" = 'wasm-bindgen 0.2.128'
cd "$root/rust"
cargo_path=${CARGO_HOME:-"$HOME/.cargo"}
RUSTFLAGS="--remap-path-prefix=$cargo_path=/cargo --remap-path-prefix=$PWD=/workspace" \
  cargo rustc --locked --release -p tmt-tui-wasm --target wasm32-unknown-unknown --crate-type cdylib,rlib
wasm_target=${CARGO_TARGET_DIR:-"$PWD/target"}
wasm-bindgen --target web --out-dir "$tmp" "$wasm_target/wasm32-unknown-unknown/release/tmt_tui_wasm.wasm"
cp "$tmp/tmt_tui_wasm_bg.wasm" "$out/tmt_tui_wasm_bg.wasm"
cp "$tmp/tmt_tui_wasm.js" "$out/tmt_tui_wasm.js"
