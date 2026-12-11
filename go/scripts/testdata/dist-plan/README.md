# Recorded CLI release manifests

Each file is a `dist-manifest.json` that a CLI release run produced from cargo-dist 0.32.0's plan,
filled by `go-dist-manifest.py`. `go-dist-plan.test.mjs` requires `go-dist-plan.py` to write each
plan exactly, field order included, apart from what the run added: the archive checksums, the
application schema and cargo-dist's `systems` (the run's cargo version and build host).

| File                                         | Source                                                     |
| -------------------------------------------- | ---------------------------------------------------------- |
| `v5.0.0-alpha.777.json`                      | release asset `dist-manifest.json` of v5.0.0-alpha.777     |
| `v5.0.0-alpha.779.json`                      | release asset `dist-manifest.json` of v5.0.0-alpha.779     |
| `v5.0.0-alpha.779-<target>.json` (three)     | artifact `native-cli-<target>-v5.0.0-alpha.779`, run 48841268031 (`<target>-dist-manifest.json`) |

Recorded with `gh release download <tag> -p dist-manifest.json` and
`gh run download 48841268031 -n native-cli-<target>-v5.0.0-alpha.779`.
