# Runtime smoke matrix

Native smoke required on full-scope PRs includes Apple Silicon (macOS 15), Linux glibc
x64 and arm64, and Linux musl x64 and arm64.

- The macOS proof requires `lipo -archs` to report exactly `arm64`.
- CI builds three raw targets once (Apple Silicon and two static musl) and reuses the musl
  executable for both Linux smokes. Preserve the `Packed install (<environment>)` check
  names and the `Native package matrix` aggregator. Each smoke runs outside the checkout
  with isolated HOME/state and no Node or Rust on the product `PATH`, and checks
  version/help, exact embedded skill bytes, managed skill installation and SQLite reopen.
- Merge groups keep the two Linux builds and four Linux smoke rows and skip the macOS
  build and install jobs (the aggregate requires `skipped` only on that event); PRs and
  native release workflows still run macOS. The queue tests each cumulative group head.
- Raw PR executables prove source-runtime behavior only, not archive inventory, notices,
  checksums or bootstrap.

For native workflow or tooling edits, select the relevant local checks below;
required CI owns the full smoke gate:

```sh
(cd typescript && corepack pnpm exec vp test run --config vitest.config.ts test/tooling/native-runtime-proof.test.ts test/tooling/verify-public-install.test.ts test/tooling/xcrun-warmup.test.ts test/tooling/release-workflow.test.ts test/tooling/ci-scope.test.ts)
(cd typescript && corepack pnpm check:tooling)
sh -n scripts/run-native-verification.sh && shellcheck scripts/run-native-verification.sh
actionlint .github/workflows/ci.yml .github/workflows/native-release-bundle.yml .github/workflows/native-release-upgrade.yml .github/workflows/native-release-smoke.yml .github/workflows/public-install-smoke-pr.yml
```

Compare job and step durations over REST against preceding runs and treat runner
queue time separately; production timings come from the next authorized pipeline release.
Preserve required job names, the merge-group macOS skip admission, cache ownership and the
`warm-xcrun` gate.
