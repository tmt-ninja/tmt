# Store from before the binary object form

Two recordings of one invented space, made once for #8424. People who used Colab before
2 November 2026 hold a store that went this way: its objects were JSON, and the step to
schema 22 rewrote them in binary. The Rust releases kept the digest of the JSON there. Do not
regenerate these with Go or edit them to make a failing test pass. CI never runs Rust.

| File | What it is | sha256 of `space.db` |
| --- | --- | --- |
| `space-21.db.gz` | As the October release left it, schema 21 | `b005649817f26b0adb88ff338bfe8c31b37207d6f5ee9732db3100c80bf8ad47` |
| `space-30.db.gz` | The same after the last Rust release upgraded it, schema 30 | `37641d6df05bbefb0e56cdb6bf4d51e3909ebbf1f1481ec02ea6f3af8ee77135` |

| Release | Archive `tmt-colab-aarch64-apple-darwin.tar.gz` | Executable |
| --- | --- | --- |
| `tmt-colab-v0.1.0-alpha.379`, commit `f6eaa1ae213f486218cc165d2d073e0c6a2ccccb` | sha256 `7ceb52464db1667c2fde63b03561348b395ee4ec23a68e21d9dba9999df86a69` | sha256 `4118cd1c7d54a9ce943ffe083d89062d2bf0bf70023fda11fc141b8ab465c069` |
| `tmt-colab-v0.1.0-alpha.653`, commit `dcf6504b5cac7ec9309e32c1a7dd8c9ba6924340` | sha256 `83d117d25756b9f152d77553ba6e5a6e066465690a57b9f164e3dfe4a35a7ec7` | sha256 `d5e7011f4b1e904d0f753f515199e128946b04bbbe1c9c9836832324fcd4f153` |

Recorded on 2026-12-20 with Core `v5.0.0-alpha.884` as `TMT_EXECUTABLE`, `env -i`, a private
`HOME` and `TMT_HOME`, and an empty `PATH`, so no tmux, browser or provider was reachable:

```sh
# alpha.379
tmt-colab page create --title 'Combined October page' --no-open --json
tmt-colab page create --title 'Plain October page' --no-open --json
tmt-colab page patch <combined> --find 'Decision for the reader' --replace 'Written in October' --json
tmt-colab page compact <combined> --json
tmt-colab page patch <combined> --find 'Which option fits?' --replace 'Added after that?' --json
# alpha.653, which upgrades the store when a serve opens it; stopped after that
tmt-colab serve --foreground --no-open --json
gzip -9n space.db
```

`owner.test-key` is the `owner.key` that Colab generated in that private `HOME`. It is a
throwaway fixture key with no other use: it was never copied from or used by a real space.
