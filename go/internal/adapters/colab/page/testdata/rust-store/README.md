# Store written by the last Rust Colab release

`space.db.gz` is a real `space.db`, recorded once for #8095. People who used a Rust
release still hold stores like it, so `TestRustWrittenStoreReads` proves that Go opens
one and reads its catalog and page. Do not regenerate it with Go or edit it to make a
failing test pass. CI never runs Rust.

| Item | Value |
| --- | --- |
| Release | `tmt-colab-v0.1.0-alpha.653`, commit `dcf6504b5cac7ec9309e32c1a7dd8c9ba6924340`; the next published release, alpha.656, is Go |
| Archive | `tmt-colab-aarch64-apple-darwin.tar.gz`, sha256 `83d117d25756b9f152d77553ba6e5a6e066465690a57b9f164e3dfe4a35a7ec7` |
| Executable | sha256 `d5e7011f4b1e904d0f753f515199e128946b04bbbe1c9c9836832324fcd4f153` |
| Core (`TMT_EXECUTABLE`) | `v5.0.0-alpha.771`, sha256 `d1a3f39479604d1402762e091410cb55c49075e624038a581fdf10716378f6c1` |
| `space.db` | sha256 `d57db5dc2f3c61d48149492f5102377f15e69e00565be50f04eb8e3bc48cfce7` |

Recorded on 2026-12-18 with `env -i`, a private `HOME` and `TMT_HOME`, and an empty
`PATH`, so no tmux, browser or provider was reachable:

```sh
tmt-colab page create --title 'Recorded page' --project Fixture --structured --no-open --json
tmt-colab block insert <page> --type paragraph --text 'Written by the last Rust release.' \
  --id 10000000-0000-4000-8000-000000000001 --json
tmt-colab page title <page> 'Renamed recorded page' --json
gzip -9n space.db
```

`owner.test-key` is the `owner.key` that Colab generated in that private `HOME`. Colab
encrypts pages under it, so the test needs it to read them. It is a throwaway fixture
key with no other use: it was never copied from or used by a real space.
