# Local native-architecture artifact proof. Not a publishing workflow.
FROM node:26.14.0-bookworm-slim@sha256:c54438ba7af5c051f986abcbd084d07111a0c442343f3c27941806a4dddcb57c AS node-tooling
RUN set -eu; corepack_dir=$(mktemp -d); trap 'rm -rf "$corepack_dir"' EXIT; \
  npm pack corepack@0.36.0 --pack-destination "$corepack_dir" --silent; \
  node -e 'const fs = require("node:fs"), crypto = require("node:crypto"); require("node:assert/strict").equal(crypto.createHash("sha512").update(fs.readFileSync(process.argv[1])).digest("base64"), "SiiJsBhZqdBiPHTEl6OT3sASrRrKIcYTQMsVGXx6EE/gM8WFMwYjeIX8Tt8RiU4Iv2J6LbT8KpGfCOsBpRWB/w==", "Corepack tarball integrity");' "$corepack_dir/corepack-0.36.0.tgz"; \
  npm install --global --ignore-scripts "$corepack_dir/corepack-0.36.0.tgz"; \
  corepack enable

FROM golang:1.27.4-bookworm@sha256:ce59b41415e2524ae99926fe1f37ce48ba8c194dcbd2a56a65436cdcefa2bd34 AS go-toolchain
FROM rust:1.97.0-bookworm@sha256:8fa55b2f3ddf97471ab6a767bfa3f37e6bad0986ba823e75fea57e2a2a5c3073 AS build
RUN apt-get update && apt-get install --no-install-recommends -y musl-tools python3 \
  && rm -rf /var/lib/apt/lists/*
RUN cargo install cargo-dist --version 0.32.0 --locked \
  && cargo install cargo-about --version 0.9.2 --locked --features cli
COPY --from=node-tooling /usr/local/bin/node /usr/local/bin/node
COPY --from=node-tooling /usr/local/lib/node_modules/corepack/ /usr/local/lib/node_modules/corepack/
RUN ln -s ../lib/node_modules/corepack/dist/corepack.js /usr/local/bin/corepack \
  && corepack enable
ARG TARGET_TRIPLE
ARG PRODUCT=cli
RUN test -n "$TARGET_TRIPLE" && rustup target add "$TARGET_TRIPLE"
WORKDIR /workspace
COPY --from=go-toolchain /usr/local/go /usr/local/go
ENV PATH="/usr/local/go/bin:${PATH}"
COPY go/go.mod go/go.sum go/VERSION go/
COPY go/cmd/ go/cmd/
COPY go/internal/ go/internal/
COPY go/scripts/go-native-artifact.sh go/scripts/go-dist-plan.py go/scripts/go-dist-manifest.py go/scripts/
COPY rust/ rust/
COPY skills/ skills/
# The Claude allowance mod setup embeds (include_bytes).
COPY drivers/claude/plugins/tmt-allowance/ drivers/claude/plugins/tmt-allowance/
# Extension skills and Cargo workspace inputs.
COPY extensions/tmt-ops/ extensions/tmt-ops/
COPY extensions/tmt-remote/rust/ extensions/tmt-remote/rust/
COPY extensions/tmt-digest/contracts/ extensions/tmt-digest/contracts/
COPY extensions/tmt-digest/pricing/ extensions/tmt-digest/pricing/
COPY extensions/tmt-colab/rust/ extensions/tmt-colab/rust/
COPY extensions/tmt-colab/contracts/ extensions/tmt-colab/contracts/
COPY extensions/tmt-digest/skills/ extensions/tmt-digest/skills/
COPY extensions/tmt-colab/skills/ extensions/tmt-colab/skills/
COPY design/tokens/tokens.json design/tokens/tokens.json
COPY design/systems/tmt-gui/generated/bundle.json design/systems/tmt-gui/generated/bundle.json
COPY design/systems/shared-attributes.json design/systems/shared-attributes.json
COPY design/systems/finding-texts.json design/systems/finding-texts.json
COPY design/browser-ui/generated/static.css design/browser-ui/generated/static.css
COPY design/browser-ui/src/shell-current-menu.css design/browser-ui/src/shell-current-menu.css
COPY design/browser-ui/generated/brand-mark-static.svg design/browser-ui/generated/brand-mark-static.svg
COPY extensions/tmt-colab/typescript/app/src/colab-header.css extensions/tmt-colab/typescript/app/src/colab-header.css
COPY extensions/tmt-colab/typescript/app/src/reader-style.css extensions/tmt-colab/typescript/app/src/reader-style.css
COPY extensions/tmt-colab/typescript/app/src/notice-card.css extensions/tmt-colab/typescript/app/src/notice-card.css
COPY extensions/tmt-colab/typescript/app/runtime-pin.json extensions/tmt-colab/typescript/app/runtime-pin.json
COPY scripts/native-cargo.sh scripts/build-native-artifact.sh scripts/
COPY dist-workspace.toml LICENSE ./
COPY typescript/package.json typescript/pnpm-lock.yaml typescript/pnpm-workspace.yaml typescript/
COPY design/browser-ui/package.json design/browser-ui/package.json
COPY contracts/ contracts/
COPY .github/components.json .github/components.json
COPY typescript/test/e2e/shard-weights.json typescript/test/e2e/shard-weights.json
COPY typescript/scripts/release-declaration.mjs typescript/scripts/release-cut-read.mjs typescript/scripts/release-upgrade.mjs typescript/scripts/ci-scope.mjs typescript/scripts/native-release-policy.mjs typescript/scripts/release-versions.mjs typescript/scripts/release-draft-assets.mjs typescript/scripts/release-source-at-ref.mjs typescript/scripts/packed-command.mjs typescript/scripts/cargo-workspace.mjs typescript/scripts/e2e-shards.mjs typescript/scripts/component-skills.mjs typescript/scripts/native-artifact-policy.mjs typescript/scripts/plan-release-builds.mjs typescript/scripts/read-stdin.mjs typescript/scripts/release-read-retry.mjs typescript/scripts/release-index.mjs typescript/scripts/
RUN cd rust && cargo fetch --locked
# A standalone extension proof consumes the same frozen snapshot as the release pipeline.
RUN --mount=type=secret,id=release-version-state \
    case "$PRODUCT" in \
      cli|driver-herdr) \
        set -eu; \
        if [ "$PRODUCT" = cli ]; then version=$(cat go/VERSION); tag=v$version; set --; \
        else version=$(cat go/cmd/tmt-driver-herdr/VERSION); tag=tmt-driver-herdr-v$version; set -- --driver-herdr; fi; \
        (cd go && go mod download); \
        go/scripts/go-native-artifact.sh "$@" "$TARGET_TRIPLE" "$version" target/distrib; \
        python3 -I go/scripts/go-dist-plan.py "$@" "$tag" "$TARGET_TRIPLE" > plan.json; \
        python3 -I go/scripts/go-dist-manifest.py plan.json target/distrib; \
        cp target/distrib/dist-manifest.json native-manifest.json; \
        mkdir -p rust/target/native-notices; \
        cp "target/distrib/$TARGET_TRIPLE-notices.txt" rust/target/native-notices/THIRD-PARTY-NOTICES.txt ;; \
      ops|digest|remote) \
        set -eu; \
        export TMT_RELEASE_VERSION_STATE=/run/secrets/release-version-state; \
        test -s "$TMT_RELEASE_VERSION_STATE"; \
        node typescript/scripts/release-declaration.mjs generate /workspace "$TMT_RELEASE_VERSION_STATE" "$PRODUCT"; \
        version=$(node -p 'JSON.parse(require("fs").readFileSync(process.env.TMT_RELEASE_VERSION_STATE, "utf8")).version'); \
        python3 -I go/scripts/go-dist-plan.py "--$PRODUCT" "tmt-$PRODUCT-v$version" "$TARGET_TRIPLE" > plan.json; \
        go/scripts/go-native-artifact.sh "--$PRODUCT" "$TARGET_TRIPLE" "$version" target/distrib; \
        python3 -I go/scripts/go-dist-manifest.py plan.json target/distrib; \
        cp target/distrib/dist-manifest.json native-manifest.json; \
        mkdir -p rust/target/native-notices; \
        cp "target/distrib/$TARGET_TRIPLE-notices.txt" rust/target/native-notices/THIRD-PARTY-NOTICES.txt; \
        cp "$TMT_RELEASE_VERSION_STATE" target/distrib/release-version-state.json ;; \
      colab) \
        test -s /run/secrets/release-version-state && \
        node typescript/scripts/release-declaration.mjs generate /workspace /run/secrets/release-version-state "$PRODUCT" && \
        TMT_RELEASE_VERSION_STATE=/run/secrets/release-version-state \
          scripts/build-native-artifact.sh "$TARGET_TRIPLE" "$PRODUCT" > native-manifest.json && \
        cp /run/secrets/release-version-state target/distrib/release-version-state.json ;; \
      *) scripts/build-native-artifact.sh "$TARGET_TRIPLE" "$PRODUCT" > native-manifest.json ;; \
    esac

FROM node-tooling AS verification
RUN apt-get update && apt-get install --no-install-recommends -y binutils \
  && rm -rf /var/lib/apt/lists/*
RUN corepack prepare pnpm@10.33.0 --activate
WORKDIR /verification
COPY go/cmd/tmt-driver-herdr/VERSION go/cmd/tmt-driver-herdr/VERSION
COPY typescript/package.json typescript/pnpm-lock.yaml typescript/pnpm-workspace.yaml typescript/
COPY design/browser-ui/package.json design/browser-ui/package.json
RUN cd typescript && pnpm --filter tmt install --frozen-lockfile --ignore-scripts
COPY .github/components.json .github/components.json
COPY typescript/test/e2e/shard-weights.json typescript/test/e2e/shard-weights.json
COPY typescript/scripts/ci-scope.mjs typescript/scripts/native-release-policy.mjs typescript/scripts/e2e-shards.mjs typescript/scripts/
COPY typescript/scripts/component-skills.mjs typescript/scripts/native-artifact-policy.mjs typescript/scripts/verify-native-artifact.mjs typescript/scripts/verify-native-installation.mjs typescript/scripts/packed-command.mjs typescript/scripts/
COPY typescript/scripts/migrated-state.mjs typescript/scripts/native-upgrade-proof.mjs typescript/scripts/native-bootstrap-proof.mjs typescript/scripts/publication-gates.mjs typescript/scripts/release-tag-refs.mjs typescript/scripts/plan-release-builds.mjs typescript/scripts/read-stdin.mjs typescript/scripts/release-cut.mjs typescript/scripts/release-draft-assets.mjs typescript/scripts/release-index.mjs typescript/scripts/release-read-retry.mjs typescript/scripts/release-source-at-ref.mjs typescript/scripts/release-versions.mjs typescript/scripts/cargo-workspace.mjs typescript/scripts/
COPY typescript/scripts/release-declaration.mjs typescript/scripts/release-cut-read.mjs typescript/scripts/release-upgrade.mjs typescript/scripts/
COPY typescript/scripts/native-runtime-proof.mjs typescript/scripts/
COPY typescript/scripts/native-install-layout.mjs typescript/scripts/native-database-layout.mjs typescript/scripts/
COPY typescript/scripts/native-application-schema.mjs typescript/scripts/
COPY typescript/test/support/performance-contract.mjs typescript/test/support/performance-contract.mjs
COPY typescript/scripts/native-bootstrap.mjs typescript/scripts/generate-native-bootstrap.mjs typescript/scripts/verify-native-bootstrap.mjs typescript/scripts/
COPY scripts/native-bootstrap.sh scripts/native-bootstrap.sh
COPY skills/tmt/SKILL.md expected-skill.md
COPY skills/tmt/SKILL.md skills/tmt/SKILL.md
COPY skills/tmt-inbox/SKILL.md skills/tmt-inbox/SKILL.md
# Compare extension archives byte for byte with their own --skills tree.
COPY extensions/tmt-digest/skills/ expected-digest-skills/
COPY extensions/tmt-ops/skills/ expected-squad-skills/
COPY --from=build /workspace/native-manifest.json ./
COPY --from=build /workspace/rust/target/native-notices/THIRD-PARTY-NOTICES.txt expected-notices.txt
COPY LICENSE expected-license.txt
COPY --from=build /workspace/target/distrib/ artifacts/
# Pass archive and target explicitly from the generator's target selection.
ENTRYPOINT ["node", "typescript/scripts/verify-native-artifact.mjs", "--manifest", "native-manifest.json", "--skill", "expected-skill.md", "--notices", "expected-notices.txt", "--license", "expected-license.txt", "--version-state", "artifacts/release-version-state.json"]
