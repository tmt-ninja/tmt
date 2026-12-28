# Installation and upgrade fixtures

Installation and upgrade sandboxes use `withReleaseSandbox` in
`typescript/test/support/native-installation.ts`. They require a real Core fixture
at the installation harness's selected `native-release-fixture/tmt` path. Build
`go/cmd/tmt` with `-tags nativecompat` and inject the shared non-publishing
preparation version through the linker. Build and place the separate Herdr
executable beside it. Run the existing version and source checks. Ordinary
process cases use the checkout's Go development build.

For a local fixture, start with a clean, committed task checkout. Use the same
synthetic version, Go linker symbol and fixture destination as the
`native-process-build` job in [`ci.yml`](../../../../.github/workflows/ci.yml). Prove the
fixture's `tmt --version` and verify that the checkout is unchanged before
running installation or upgrade tests. Keep the fixture private and never
publish its version.

## Process fixture builds

Build the Go CLI and Herdr independently. The process job may receive these as
verified same-run artifacts. Extension archive cases also need `tmt-ops`,
`tmt-remote`, `tmt-page` and `tmt-digest` for the selected scenarios.
Build the Pages verifier peer on the host before the tooling tests:

```sh
(cd go && CGO_ENABLED=0 go build -trimpath -tags nativecompat -o bin/fixtures/colab-runtime-fixture ./test/fixtures/colab-runtime-fixture)
```

Use an absolute `TMT_TEST_COLAB_FIXTURE` for a different output path.

## Synthetic preparation version

Non-publishing `prepare` rehearsals and installation fixtures use
`<committed major.minor.patch>-alpha.999999`, derived only through
`release-versions.syntheticAlphaVersion`. This synthetic version is never a real
cut or publication target. Preparation keeps the draft tag empty, creates no Git
tag and runs all source, archive and installation gates against the injected
version. It adds no dispatch input and activates no product.

## Development version comparisons

The infra tooling comparer, `typescript/scripts/release-versions.mjs::compareVersions`,
orders exact `X.Y.Z-dev` below every non-dev version with the same major, minor and
patch. Numeric core-version precedence and ordering between non-dev versions retain
Semantic Versioning rules. Other prerelease identifiers, including `dev.1`, keep
their ordinary semver ordering.

This comparison rule does not make dev builds eligible for installation or
publication. Native release channels and managed receipts accept only their
release versions; installation fixtures still use the injected synthetic alpha
above. Skill drift compares content and owned links, and companion probes compare
exact versions; neither uses release precedence.

## Native recording driver

Extension-upgrade proofs use one native recording driver on macOS and Linux.
Build it before running `test/native/extension-upgrade-proof.test.ts`:

```sh
(cd go && CGO_ENABLED=0 go build -trimpath -tags nativecompat -o bin/fixtures/recording-cli-fixture ./test/fixtures/recording-cli-fixture)
(cd typescript && corepack pnpm exec vp test run --config test/native/vitest.config.ts test/native/extension-upgrade-proof.test.ts)
```

The driver is selected from `go/bin/fixtures/recording-cli-fixture`,
matching the host architecture.
Build it for any selected native extension-upgrade proof. The synthetic driver archive's
`NATIVE-INSTALL.md` contains JSON with absolute `executable` and `log` fixture
paths; the driver records the first two arguments and replaces itself with the
selected CLI, preserving argv, stdio, cwd, environment and exit behavior.
The note is fixture configuration, not shipped installation guidance.
Publish the built bytes through `writeExecutable`; do not package a shell driver,
compile during a scenario, relax exact Mach-O inspection or extend its deadline.
