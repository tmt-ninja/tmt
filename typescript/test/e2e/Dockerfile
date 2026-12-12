FROM rust:1.97.0-bookworm@sha256:8fa55b2f3ddf97471ab6a767bfa3f37e6bad0986ba823e75fea57e2a2a5c3073 AS native-tests
WORKDIR /native/rust
COPY rust/ ./
COPY drivers/herdr/rust/ ../drivers/herdr/rust/
COPY skills/ ../skills/
# The Claude allowance mod setup embeds (include_bytes).
COPY drivers/claude/plugins/tmt-allowance/ ../drivers/claude/plugins/tmt-allowance/
# The squad extension: built for its E2E scenarios.
COPY extensions/tmt-ops/ ../extensions/tmt-ops/
COPY extensions/tmt-remote/rust/ ../extensions/tmt-remote/rust/
COPY extensions/tmt-digest/rust/ ../extensions/tmt-digest/rust/
COPY extensions/tmt-digest/contracts/ ../extensions/tmt-digest/contracts/
COPY extensions/tmt-digest/pricing/ ../extensions/tmt-digest/pricing/
COPY extensions/tmt-colab/rust/ ../extensions/tmt-colab/rust/
COPY extensions/tmt-colab/contracts/ ../extensions/tmt-colab/contracts/
COPY extensions/tmt-digest/skills/ ../extensions/tmt-digest/skills/
COPY extensions/tmt-colab/skills/ ../extensions/tmt-colab/skills/
COPY design/tokens/tokens.json ../design/tokens/tokens.json
COPY design/systems/tmt-gui/generated/bundle.json ../design/systems/tmt-gui/generated/bundle.json
COPY design/systems/shared-attributes.json ../design/systems/shared-attributes.json
COPY design/systems/finding-texts.json ../design/systems/finding-texts.json
COPY design/browser-ui/generated/static.css ../design/browser-ui/generated/static.css
COPY design/browser-ui/src/shell-current-menu.css ../design/browser-ui/src/shell-current-menu.css
COPY design/browser-ui/generated/brand-mark-static.svg ../design/browser-ui/generated/brand-mark-static.svg
COPY extensions/tmt-colab/typescript/app/src/colab-header.css ../extensions/tmt-colab/typescript/app/src/colab-header.css
COPY extensions/tmt-colab/typescript/app/src/reader-style.css ../extensions/tmt-colab/typescript/app/src/reader-style.css
COPY extensions/tmt-colab/typescript/app/src/notice-card.css ../extensions/tmt-colab/typescript/app/src/notice-card.css
COPY extensions/tmt-colab/typescript/app/runtime-pin.json ../extensions/tmt-colab/typescript/app/runtime-pin.json
COPY extensions/tmt-colab/typescript/app/terminal-frame-assets/tmt_tui_wasm_bg.wasm ../extensions/tmt-colab/typescript/app/terminal-frame-assets/tmt_tui_wasm_bg.wasm
COPY contracts/ ../contracts/
ARG TMT_NATIVE_PROFILE=dev
# Every cargo command below reads this; `pnpm test:e2e` forwards a host value.
ARG CARGO_BUILD_JOBS=default
# 1 also compiles tmt-cli in this image, only for go.yml's mixed SQLite peer and synthetic alpha
# fixture steps, which build it again offline here until they move off Rust (#6938). The native
# parity arm runs the pinned release from the native-cli stage below, never this build.
# ci.yml's Docker E2E tests the Go tmt and leaves it 0.
ARG TMT_E2E_NATIVE_CLI=0
# The example build is package-scoped like the dependency archive's cook (dependency-cache.Dockerfile): an unscoped
# example build resolves features across the workspace and rebuilds archived dependencies.
ENV CARGO_PROFILE_DEV_DEBUG=0 CARGO_INCREMENTAL=0
RUN case "$TMT_NATIVE_PROFILE" in dev) native_output=debug ;; release) native_output=release ;; *) exit 2 ;; esac \
  && cargo build --locked --example tmux-probe -p tmt-adapters \
  && cargo build --locked --profile "$TMT_NATIVE_PROFILE" -p tmt-ops \
  && cargo build --locked --profile "$TMT_NATIVE_PROFILE" -p tmt-remote \
  && mkdir -p /native-artifacts \
  && if [ "$TMT_E2E_NATIVE_CLI" = 1 ]; then \
    cargo build --locked --profile "$TMT_NATIVE_PROFILE" -p tmt-cli; \
  fi \
  && cp target/debug/examples/tmux-probe /native-artifacts/tmux-probe \
  && cp "target/$native_output/tmt-ops" /native-artifacts/tmt-ops \
  && cp "target/$native_output/tmt-remote" /native-artifacts/tmt-remote
# Keep the shared build layer independent of this shard-only selection.
ARG TMT_E2E_ADAPTER_TESTS=1
RUN if [ "$TMT_E2E_ADAPTER_TESTS" = 0 ]; then \
    echo "Skipping tmt-adapters test compile (TMT_E2E_ADAPTER_TESTS=0)"; \
    touch /native-artifacts/adapter-tests; \
  else \
    cargo test --locked --no-run -p tmt-adapters \
      && find target/debug/deps -maxdepth 1 -type f -name 'tmt_adapters-*' -executable \
        -exec cp {} /native-artifacts/adapter-tests ';'; \
  fi

# 1 adds the pinned published Rust CLI, only for go.yml's native parity arm (#6938, phase 2).
# ci.yml's Docker E2E tests the Go tmt and leaves it 0. The pins file owns the release and its
# sha256; the script refuses an archive whose digest differs before extracting it.
FROM native-tests AS native-cli
ARG TMT_E2E_NATIVE_CLI=0
COPY go/scripts/native-release-oracle.sh ../go/scripts/native-release-oracle.sh
COPY go/test/parity/native-release.pins ../go/test/parity/native-release.pins
RUN mkdir /native-cli && if [ "$TMT_E2E_NATIVE_CLI" = 1 ]; then \
    tmt=$(sh ../go/scripts/native-release-oracle.sh /native-release) \
      && cp "$tmt" /native-cli/tmt && /native-cli/tmt --version; \
  fi

# The shipped CLI is the Go tmt (#6938), built at go/VERSION into its Go-owned path.
FROM golang:1.27.4-bookworm@sha256:ce59b41415e2524ae99926fe1f37ce48ba8c194dcbd2a56a65436cdcefa2bd34 AS go-cli
WORKDIR /src/go
COPY go/go.mod go/go.sum ./
RUN go mod download
COPY go/cmd/ ./cmd/
COPY go/internal/ ./internal/
COPY go/scripts/build-cli.sh ./scripts/build-cli.sh
COPY go/VERSION ./VERSION
RUN sh scripts/build-cli.sh /go-cli/tmt

FROM go-cli AS go-fixtures
COPY go/test/fixtures/ ./test/fixtures/
RUN mkdir -p /go-fixtures \
  && CGO_ENABLED=0 go build -trimpath -tags nativecompat -o /go-fixtures/ \
    ./test/fixtures/runtime-caller-fixture ./test/fixtures/claude-hook-fixture \
    ./test/fixtures/codex-channel-fixture

FROM node:26.14.0-bookworm-slim@sha256:c54438ba7af5c051f986abcbd084d07111a0c442343f3c27941806a4dddcb57c
RUN set -eu; corepack_dir=$(mktemp -d); trap 'rm -rf "$corepack_dir"' EXIT; \
  npm pack corepack@0.36.0 --pack-destination "$corepack_dir" --silent; \
  node -e 'const fs = require("node:fs"), crypto = require("node:crypto"); require("node:assert/strict").equal(crypto.createHash("sha512").update(fs.readFileSync(process.argv[1])).digest("base64"), "SiiJsBhZqdBiPHTEl6OT3sASrRrKIcYTQMsVGXx6EE/gM8WFMwYjeIX8Tt8RiU4Iv2J6LbT8KpGfCOsBpRWB/w==", "Corepack tarball integrity");' "$corepack_dir/corepack-0.36.0.tgz"; \
  npm install --global --ignore-scripts "$corepack_dir/corepack-0.36.0.tgz"; \
  corepack enable
ARG TMUX_VERSION=3.3a-3
ARG PROCPS_VERSION=2:4.0.2-3
RUN apt-get update \
  && apt-get install --no-install-recommends -y "tmux=${TMUX_VERSION}" "procps=${PROCPS_VERSION}" bash-completion zsh fish python3 make g++ \
  && rm -rf /var/lib/apt/lists/*
RUN corepack prepare pnpm@10.33.0 --activate
WORKDIR /workspace
COPY typescript/package.json typescript/pnpm-lock.yaml typescript/pnpm-workspace.yaml typescript/
COPY design/browser-ui/package.json design/browser-ui/package.json
RUN cd typescript && pnpm --filter tmt install --frozen-lockfile
COPY . .
# The Rust adapter suite still selects the Rust probe for its command-shape assertions (#7462).
COPY --from=native-tests /native-artifacts/tmux-probe /opt/tmt-tests/tmux-probe
COPY --from=go-fixtures /go-fixtures/runtime-caller-fixture /opt/tmt-tests/codex
COPY --from=go-fixtures /go-fixtures/codex-channel-fixture /opt/tmt-tests/codex-channel-fixture
COPY --from=go-fixtures /go-fixtures/claude-hook-fixture /opt/tmt-tests/claude
COPY --from=go-fixtures /go-fixtures/claude-hook-fixture /opt/tmt-tests/hook-runtime/codex
COPY --from=native-tests /native-artifacts/adapter-tests /opt/tmt-tests/adapter-tests
# Exercise the same unset-selector path as a developer checkout: the default
# CLI is the Go tmt at go/bin/tmt; the extension fixtures stay Cargo outputs.
COPY --from=go-cli /go-cli/tmt /workspace/go/bin/tmt
# Empty unless TMT_E2E_NATIVE_CLI=1: the pinned Rust release at its native developer path.
COPY --from=native-cli /native-cli/ /workspace/rust/target/debug/
# Ops suites find the Ops companion beside the selected CLI, as in a release.
COPY --from=native-tests /native-artifacts/tmt-ops /workspace/go/bin/tmt-ops
COPY --from=native-tests /native-artifacts/tmt-ops /workspace/rust/target/debug/tmt-ops
COPY --from=native-tests /native-artifacts/tmt-remote /workspace/rust/target/debug/tmt-remote
# test/support/cli-process launches native scenarios through this neutral caller fixture.
COPY --from=go-fixtures /go-fixtures/runtime-caller-fixture /workspace/go/bin/fixtures/runtime-caller-fixture
# Selection changes never invalidate the Cargo or frozen-pnpm build layers above.
COPY typescript/scripts/e2e-adapter-tests.mjs /opt/tmt-tests/e2e-adapter-tests.mjs
ENV TMT_TEST_TMUX_PROBE='{"executable":"/opt/tmt-tests/tmux-probe","args":[]}'
# Run process lifecycle tests under the wrapper's --init, not a build-stage
# shell that may retain orphan zombies. Both suites share network isolation.
# TMT_E2E_FILES (validated plain file names) limits the suite to those files, and
# TMT_E2E_ADAPTER_TESTS=0 skips the pinned-ps adapter slice; CI sets both per shard. Vitest
# matches a positional filter by substring, so each name becomes the anchored path
# test/e2e/<name>: a bare routing.e2e.test.ts would also select check-routing.e2e.test.ts.
CMD ["sh", "-c", "if [ \"${TMT_E2E_ADAPTER_TESTS:-1}\" = 1 ]; then node /opt/tmt-tests/e2e-adapter-tests.mjs; fi && cd /workspace/typescript && for name in $TMT_E2E_FILES; do set -- \"$@\" \"test/e2e/$name\"; done && exec pnpm exec vp test run --config test/e2e/vitest.config.ts \"$@\""]
