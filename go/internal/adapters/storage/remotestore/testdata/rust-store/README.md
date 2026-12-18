# Store written by the last Rust Remote release

`remote.db.gz` is a real `remote.db`, recorded once for #8095. People who used a
Rust release still hold stores like it, so `TestRustWrittenStoreOpens` proves that
Go opens one and keeps its machine, paired device and member. Do not regenerate it
with Go or edit it to make a failing test pass. CI never runs Rust.

| Item | Value |
| --- | --- |
| Release | `tmt-remote-v0.1.0-alpha.400`, commit `32224d707a2791beb0129312a38e9aaf70633696`; the next published release, alpha.401, is Go |
| Archive | `tmt-remote-aarch64-apple-darwin.tar.gz`, sha256 `21e7376de6df30787d0ec11e5ed760011a059395f02a292d6c46f1464eefdee6` |
| Executable | sha256 `0546ac202ac1b541eb6ec80d79916160df52ace3ea651d48c67272b79880bc9f` |
| Core (`TMT_EXECUTABLE`) | `v5.0.0-alpha.771`, sha256 `d1a3f39479604d1402762e091410cb55c49075e624038a581fdf10716378f6c1` |
| `remote.db` | sha256 `87bd3d0a8ed5cf5685e57f8112e880a2be9c5eb5ad0b304f9d5a812ee6818011` |

Recorded on 2026-12-18 with `env -i`, a private `HOME` and `TMT_HOME`, and an empty
`PATH`, so no tmux, browser or provider was reachable:

```sh
tmt-remote settings remote-name 'Recorded remote' --json
tmt-remote serve --background --port 0 --json
tmt-remote pair --json --no-open --name 'Recorded device' # confirmed on stdin
tmt-remote stop --json
gzip -9n remote.db
```

The paired device was `pair()` from `remote-client/src/device.ts`, run in Node with a
key that was never saved. The machine's private key is not part of the fixture.
